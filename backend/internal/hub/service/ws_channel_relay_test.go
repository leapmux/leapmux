package service

import (
	"context"
	"encoding/binary"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/sendq"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/coder/websocket"
	"github.com/leapmux/leapmux/channelwire"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/channelmgr"
	"github.com/leapmux/leapmux/internal/hub/oauthapp"
	"github.com/leapmux/leapmux/internal/hub/store"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/hub/workermgr"
	"github.com/leapmux/leapmux/internal/hub/workermgr/workermgrtest"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/workerkeys/workerkeystest"
)

func newTestAuthContexts(t *testing.T) *auth.AuthContextRegistry {
	t.Helper()
	_, registry := hubtestutil.NewAuthInterceptor(t, auth.InterceptorOptions{SessionHasher: hubtestutil.TestSecretHasher()})
	t.Cleanup(registry.Stop)
	return registry
}

// insecureCookies is the secure-cookie answer these relay tests run
// under: plain HTTP test servers, where the __Host- cookie name would be
// wrong.
func insecureCookies(context.Context) bool { return false }

func TestWebSocketHandlersRequireAuthContextRegistry(t *testing.T) {
	t.Parallel()

	assert.Panics(t, func() {
		NewChannelRelayHandler(nil, hubtestutil.TestSecretHasher(), newTestRegistry(), nil, nil, nil, insecureCookies, sendq.NewMaxBytesPoolForTest())
	})
	assert.Panics(t, func() {
		NewUserEventsHandler(nil, hubtestutil.TestSecretHasher(), nil, nil, nil, nil, insecureCookies, sendq.NewMaxBytesPoolForTest())
	})
}

// TestUserEventsHandlerRequiresQueuePool pins the same gate on the OTHER
// required dependency. Without a pool the subscriber queues would be the one
// outbound path in the Hub with no memory bound -- the state issue #361 exists
// to end -- and it would surface as a slow leak nobody attributes rather than
// as a startup failure.
func TestUserEventsHandlerRequiresQueuePool(t *testing.T) {
	t.Parallel()

	assert.Panics(t, func() {
		NewUserEventsHandler(nil, hubtestutil.TestSecretHasher(), nil, nil, newTestAuthContexts(t), nil, insecureCookies, nil)
	})
}

// TestChannelRelayHandlerRequiresWorkerRegistry pins the OTHER dependency the
// relay constructor refuses. A nil *workermgr.Manager is not catchable by the
// close dispatcher that receives it -- narrowed to a one-method interface, a
// nil pointer becomes a NON-nil interface value -- so without this guard the
// first channel teardown panics on a nil receiver, on the caller's goroutine,
// long after startup. Several tests in this file used to pass nil here.
func TestChannelRelayHandlerRequiresWorkerRegistry(t *testing.T) {
	t.Parallel()

	assert.Panics(t, func() {
		NewChannelRelayHandler(nil, hubtestutil.TestSecretHasher(), nil, nil, newTestAuthContexts(t), nil, insecureCookies, sendq.NewMaxBytesPoolForTest())
	})
}

// newTestRegistry is a real registry with no user-directed reach, for tests
// that exercise the relay's auth paths rather than worker delivery.
func newTestRegistry() *workermgr.Manager {
	return workermgr.New(workermgr.DenyAllReach())
}

// TestWSReadLimit_AcceptsLargeChunk verifies that a WebSocket connection with
// SetReadLimit(WSReadLimit) accepts messages up to the maximum chunk size
// (maxChunkCiphertext + framing overhead), which would fail with the library's
// default 32KB limit.
func TestWSReadLimit_AcceptsLargeChunk(t *testing.T) {
	t.Parallel()

	// Build a ChannelMessage whose wire format (4-byte length prefix +
	// protobuf) exceeds the default 32KB WebSocket read limit.
	// Use 64KB of ciphertext — the maximum single Noise transport message.
	ciphertext := []byte(strings.Repeat("X", 65535))
	msg := &leapmuxv1.ChannelMessage{
		ChannelId:  "test-channel",
		Ciphertext: ciphertext,
	}

	data, err := proto.Marshal(msg)
	require.NoError(t, err)

	frame := make([]byte, 4+len(data))
	binary.BigEndian.PutUint32(frame[:4], uint32(len(data)))
	copy(frame[4:], data)

	// Sanity: the frame must exceed the default 32KB read limit.
	require.Greater(t, len(frame), 32768, "test frame must exceed default WS read limit")

	// Start a test server that reads one message using the relay's read limit.
	received := make(chan *leapmuxv1.ChannelMessage, 1)
	readErr := make(chan error, 1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			readErr <- err
			return
		}
		defer func() { _ = ws.Close(websocket.StatusNormalClosure, "") }()

		ws.SetReadLimit(channelwire.WSReadLimit)

		got, rerr := channelwire.ReadChannelMessage(r.Context(), ws)
		if rerr != nil {
			readErr <- rerr
			return
		}
		received <- got
	}))
	defer srv.Close()

	// Connect and send the large message.
	ctx := context.Background()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	ws, _, err := websocket.Dial(ctx, wsURL, nil)
	require.NoError(t, err)
	defer func() { _ = ws.Close(websocket.StatusNormalClosure, "") }()

	// Send the frame that exceeds the server's default read limit.
	err = ws.Write(ctx, websocket.MessageBinary, frame)
	require.NoError(t, err)

	select {
	case got := <-received:
		assert.Equal(t, msg.GetChannelId(), got.GetChannelId())
		assert.Len(t, got.GetCiphertext(), len(msg.GetCiphertext()))
	case rerr := <-readErr:
		t.Fatalf("server read failed: %v", rerr)
	}
}

func TestChannelRelay_NoCookie_Returns401(t *testing.T) {
	t.Parallel()

	handler := NewChannelRelayHandler(nil, hubtestutil.TestSecretHasher(), newTestRegistry(), nil, newTestAuthContexts(t), nil, insecureCookies, sendq.NewMaxBytesPoolForTest())

	req := httptest.NewRequest(http.MethodGet, "/ws/channel", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Equal(t, "unauthorized\n", rec.Body.String())
}

type httpAuthFailureStore struct{ store.Store }

func (httpAuthFailureStore) Sessions() store.SessionStore {
	return httpAuthFailureSessions{}
}

type httpAuthFailureSessions struct{ store.SessionStore }

func (httpAuthFailureSessions) ValidateWithUser(context.Context, string, time.Time) (*store.SessionWithUser, error) {
	return nil, errors.New("sensitive database failure")
}

func TestWebSocketHandlers_InternalAuthFailureReturnsGeneric500(t *testing.T) {
	t.Parallel()

	handlers := map[string]http.Handler{
		"channel relay": NewChannelRelayHandler(httpAuthFailureStore{}, hubtestutil.TestSecretHasher(), newTestRegistry(), nil, newTestAuthContexts(t), nil, insecureCookies, sendq.NewMaxBytesPoolForTest()),
		"user events":   NewUserEventsHandler(httpAuthFailureStore{}, hubtestutil.TestSecretHasher(), nil, nil, newTestAuthContexts(t), nil, insecureCookies, sendq.NewMaxBytesPoolForTest()),
	}
	for name, handler := range handlers {
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/ws", nil)
			req.AddCookie(auth.BuildSessionCookie(auth.FormatSessionToken(strings.Repeat("i", 48), strings.Repeat("s", 48)), time.Now().Add(time.Hour), false))
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			assert.Equal(t, http.StatusInternalServerError, rec.Code)
			assert.Equal(t, "internal server error\n", rec.Body.String())
		})
	}
}

func TestChannelRelay_SubprotocolToken_NotAccepted(t *testing.T) {
	t.Parallel()

	handler := NewChannelRelayHandler(nil, hubtestutil.TestSecretHasher(), newTestRegistry(), nil, newTestAuthContexts(t), nil, insecureCookies, sendq.NewMaxBytesPoolForTest())

	req := httptest.NewRequest(http.MethodGet, "/ws/channel", nil)
	req.Header.Set("Sec-WebSocket-Protocol", "channel-relay, auth.token.some-token")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	// Should still fail — subprotocol auth is no longer accepted.
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

// TestWSReadLimit_DefaultRejectsLargeChunk verifies that without SetReadLimit,
// the default 32KB limit causes a read failure for large messages. This
// confirms the fix is actually necessary.
func TestWSReadLimit_DefaultRejectsLargeChunk(t *testing.T) {
	t.Parallel()

	ciphertext := []byte(strings.Repeat("X", 65535))
	msg := &leapmuxv1.ChannelMessage{
		ChannelId:  "test-channel",
		Ciphertext: ciphertext,
	}

	data, err := proto.Marshal(msg)
	require.NoError(t, err)

	frame := make([]byte, 4+len(data))
	binary.BigEndian.PutUint32(frame[:4], uint32(len(data)))
	copy(frame[4:], data)

	// Server does NOT call SetReadLimit — uses library default (32KB).
	readErr := make(chan error, 1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			readErr <- err
			return
		}
		defer func() { _ = ws.Close(websocket.StatusNormalClosure, "") }()

		// No SetReadLimit — default applies.
		_, rerr := channelwire.ReadChannelMessage(r.Context(), ws)
		readErr <- rerr
	}))
	defer srv.Close()

	ctx := context.Background()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	ws, _, err := websocket.Dial(ctx, wsURL, nil)
	require.NoError(t, err)
	defer func() { _ = ws.Close(websocket.StatusNormalClosure, "") }()

	err = ws.Write(ctx, websocket.MessageBinary, frame)
	require.NoError(t, err)

	rerr := <-readErr
	require.Error(t, rerr, "default read limit should reject large messages")
}

// --- Bearer authentication on the WebSocket upgrade ---
//
// The relay accepts three auth modes: solo, cookie, Bearer. The cookie
// path is exercised indirectly by every workspace test in this package
// already; these tests pin down the Bearer path that the leapmux control
// CLI relies on. Solo mode is covered by the smoke test below to keep
// the matrix complete in one place.

// newBearerRelay returns a ChannelRelayHandler with a real
// TokenValidator wired in, plus the store handle the test uses to
// seed api_token rows directly. The relay's ServeHTTP exits early
// before BindUser when authentication fails, so the workermgr/
// channelmgr arguments stay nil — they're never reached on the
// rejection paths.
func newBearerRelay(t *testing.T) (*ChannelRelayHandler, store.Store, *auth.TokenValidator) {
	t.Helper()
	st := hubtestutil.OpenTestStore(t)
	hubtestutil.CreateTestAdmin(t, st)
	tv, err := auth.NewTokenValidator(st, []byte("0123456789abcdef0123456789abcdef"))
	require.NoError(t, err)
	h := NewChannelRelayHandler(st, hubtestutil.TestSecretHasher(), newTestRegistry(), nil, newTestAuthContexts(t), nil, insecureCookies, sendq.NewMaxBytesPoolForTest()).WithTokenValidator(tv)
	return h, st, tv
}

// mintAdminAPIToken mints the CLI's default grant: everything except admin:*.
// See mintScopedAPIToken for an arbitrary one.
func mintAdminAPIToken(t *testing.T, st store.Store, tv *auth.TokenValidator) string {
	t.Helper()
	return mintScopedAPIToken(t, st, tv, authscope.NonAdminGrant().String())
}

// Calling /ws/channel without WebSocket-upgrade headers makes the
// upgrade fail at the http layer. We assert just the auth gate by
// hitting the handler with an httptest.NewRecorder, which lets us
// observe the auth error before the upgrade attempt.
func TestChannelRelay_Bearer_RejectsUnknownToken(t *testing.T) {
	t.Parallel()

	h, _, _ := newBearerRelay(t)
	req := httptest.NewRequest(http.MethodGet, "/ws/channel", nil)
	req.Header.Set("Authorization", "Bearer lmx_unknown_id_unknown_secret")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestChannelRelay_Bearer_RejectsRevokedToken(t *testing.T) {
	t.Parallel()

	h, st, tv := newBearerRelay(t)
	bearer := mintAdminAPIToken(t, st, tv)
	// Pull the token id out of "lmx_<kind><id>_<secret>" — strip
	// the prefix, drop the kind char, then take everything before
	// the next underscore.
	rest := strings.TrimPrefix(bearer, "lmx_")
	rest = rest[1:] // skip kind char
	tokenID := rest[:strings.Index(rest, "_")]
	_, err := st.APITokens().Revoke(context.Background(), tokenID)
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodGet, "/ws/channel", nil)
	req.Header.Set("Authorization", "Bearer "+bearer)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestChannelRelay_Bearer_RejectsExpiredToken(t *testing.T) {
	t.Parallel()

	h, st, tv := newBearerRelay(t)
	u, err := st.Users().GetByUsername(context.Background(), "admin")
	require.NoError(t, err)
	tokenID := id.Generate()
	secret := auth.MintAccessSecret()
	past := time.Now().Add(-time.Minute)
	require.NoError(t, st.APITokens().Create(context.Background(), store.CreateAPITokenParams{
		Issuance: store.APITokenIssuanceAuthorizationCode,
		ID:       tokenID, UserID: userid.MustNew(u.ID), ClientID: oauthapp.ControlCLIClientID, InstallationName: "test", GrantedScopes: authscope.NonAdminGrant().String(),
		SecretHash: tv.HashSecret(secret), ExpiresAt: &past,
	}))

	req := httptest.NewRequest(http.MethodGet, "/ws/channel", nil)
	req.Header.Set("Authorization", "Bearer "+auth.FormatBearer(auth.BearerKindAPI, tokenID, secret))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestChannelRelay_Bearer_RejectsMalformedBearer(t *testing.T) {
	t.Parallel()

	h, _, _ := newBearerRelay(t)
	for _, header := range []string{
		"Bearer lmx_no_underscore_in_secret",
		"Bearer lmx__missing_id",
		"Bearer not-a-bearer",
		"Token lmx_some_thing", // wrong scheme
	} {
		req := httptest.NewRequest(http.MethodGet, "/ws/channel", nil)
		req.Header.Set("Authorization", header)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusUnauthorized, rec.Code, "header=%q should be rejected", header)
	}
}

func TestChannelRelay_Bearer_RejectsWhenValidatorNotWired(t *testing.T) {
	t.Parallel()

	// Without WithTokenValidator, the relay must reject lmx_* bearers
	// rather than fall through to the cookie path or panic. This
	// matches the deployed shape where bearer support is a deliberate
	// opt-in for the multi-user-hub.
	st := hubtestutil.OpenTestStore(t)
	hubtestutil.CreateTestAdmin(t, st)
	h := NewChannelRelayHandler(st, hubtestutil.TestSecretHasher(), newTestRegistry(), nil, newTestAuthContexts(t), nil, insecureCookies, sendq.NewMaxBytesPoolForTest())

	req := httptest.NewRequest(http.MethodGet, "/ws/channel", nil)
	req.Header.Set("Authorization", "Bearer lmx_anything_anything")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestChannelRelay_Bearer_AcceptsValidToken(t *testing.T) {
	t.Parallel()

	// Spin up a real httptest.Server with the relay so the WebSocket
	// upgrade can complete and BindUser actually runs. Wire real
	// (empty) channelmgr/workermgr instances so we never trip a nil
	// pointer panic on the success path.
	st := hubtestutil.OpenTestStore(t)
	hubtestutil.CreateTestAdmin(t, st)
	tv, err := auth.NewTokenValidator(st, []byte("0123456789abcdef0123456789abcdef"))
	require.NoError(t, err)

	cm := channelmgr.New(0)
	wm := workermgr.New(workermgr.DenyAllReach())
	h := NewChannelRelayHandler(st, hubtestutil.TestSecretHasher(), wm, cm, newTestAuthContexts(t), nil, insecureCookies, sendq.NewMaxBytesPoolForTest()).WithTokenValidator(tv)

	bearer := mintAdminAPIToken(t, st, tv)

	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/channel"
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+bearer)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPHeader: hdr})
	require.NoError(t, err, "valid bearer must complete the WebSocket upgrade")
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()
}

func TestChannelRelay_BearerRevocationClosesLiveConnection(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	hubtestutil.CreateTestAdmin(t, st)
	tv, err := auth.NewTokenValidator(st, []byte("0123456789abcdef0123456789abcdef"))
	require.NoError(t, err)
	_, cache := hubtestutil.NewAuthInterceptor(t, auth.InterceptorOptions{SessionHasher: hubtestutil.TestSecretHasher(), Store: st, TokenValidator: tv})
	t.Cleanup(cache.Stop)

	cm := channelmgr.New(0)
	wm := workermgr.New(workermgr.DenyAllReach())
	handler := NewChannelRelayHandler(st, hubtestutil.TestSecretHasher(), wm, cm, cache, nil, insecureCookies, sendq.NewMaxBytesPoolForTest()).
		WithTokenValidator(tv)
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	bearer := mintAdminAPIToken(t, st, tv)
	kind, tokenID, _, err := auth.ParseBearer(bearer)
	require.NoError(t, err)
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+bearer)
	conn, _, err := websocket.Dial(context.Background(), "ws"+strings.TrimPrefix(srv.URL, "http")+"/ws/channel", &websocket.DialOptions{
		HTTPHeader: hdr,
	})
	require.NoError(t, err)
	defer func() { _ = conn.CloseNow() }()

	cache.EvictBearer(auth.NewBearerRef(kind, tokenID))
	readCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, _, err = conn.Read(readCtx)
	require.Error(t, err, "revoking the authenticating bearer must close the upgraded relay")
	require.NotErrorIs(t, err, context.DeadlineExceeded,
		"the relay remained open after its authenticated lease was cancelled")
}

// delegationRelayFixture is a user, a Worker of that user, and a delegation
// bearer scoped to that Worker, for a test that relays through /ws/channel.
type delegationRelayFixture struct {
	st       store.Store
	tv       *auth.TokenValidator
	userID   string
	workerID string
	bearer   string
	// authInfo is the AuthInfo of a channel that the bearer opened, so the relay
	// lets the bearer's connection use it.
	authInfo channelmgr.AuthInfo
}

func newDelegationRelayFixture(t *testing.T) delegationRelayFixture {
	t.Helper()
	st := hubtestutil.OpenTestStore(t)
	tv, err := auth.NewTokenValidator(st, []byte("0123456789abcdef0123456789abcdef"))
	require.NoError(t, err)

	userID := id.Generate()
	require.NoError(t, st.Users().Create(context.Background(), store.CreateUserParams{
		ID: userID, Username: "relay-user-" + id.Generate()[:6],
	}))
	workspaceID := id.Generate()
	require.NoError(t, st.Workspaces().Create(context.Background(), store.CreateWorkspaceParams{
		ID: workspaceID, OwnerUserID: userid.MustNew(userID), RootNodeID: id.Generate(),
	}))
	workerID := id.Generate()
	require.NoError(t, st.Workers().Create(context.Background(), store.CreateWorkerParams{
		ID:            workerID,
		AuthTokenHash: hubtestutil.TestSecretHasher().Hash(id.Generate()),
		RegisteredBy:  userid.MustNew(userID),
		PublicKeys:    store.WorkerPublicKeysFromProto(workerkeystest.Keys(workerkeystest.SeededWorkerFill)),
	}))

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
	return delegationRelayFixture{
		st:       st,
		tv:       tv,
		userID:   userID,
		workerID: workerID,
		bearer:   auth.FormatBearer(auth.BearerKindDelegation, tokenID, secret),
		authInfo: channelmgr.AuthInfo{Credential: auth.DelegationCredential(tokenID, workerID)},
	}
}

// dial opens /ws/channel on srv with the fixture's bearer.
func (f delegationRelayFixture) dial(ctx context.Context, t *testing.T, srv *httptest.Server) *websocket.Conn {
	t.Helper()
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+f.bearer)
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/ws/channel",
		&websocket.DialOptions{HTTPHeader: hdr})
	require.NoError(t, err)
	return conn
}

func TestChannelRelay_DelegationCannotAttachUnscopedChannel(t *testing.T) {
	t.Parallel()

	fx := newDelegationRelayFixture(t)
	workerID := fx.workerID

	cm := channelmgr.New(0)
	wm := workermgr.New(workermgr.DenyAllReach())
	unscopedChannelID := id.Generate()
	scopedChannelID := id.Generate()
	cm.RegisterForWorkerConn(unscopedChannelID, workerID, 0, fx.userID, channelmgr.AuthInfo{}, nil)
	cm.RegisterForWorkerConn(scopedChannelID, workerID, 0, fx.userID, fx.authInfo, nil)

	workerMsgs := make(chan *leapmuxv1.ConnectResponse, 4)
	wconn := workermgrtest.NewConnWithWrite(t, workerID, func(msg *leapmuxv1.ConnectResponse) error {
		workerMsgs <- msg
		return nil
	})
	_, _ = wm.Register(wconn)

	srv := httptest.NewServer(NewChannelRelayHandler(fx.st, hubtestutil.TestSecretHasher(), wm, cm, newTestAuthContexts(t), nil, insecureCookies, sendq.NewMaxBytesPoolForTest()).WithTokenValidator(fx.tv))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	conn := fx.dial(ctx, t, srv)
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()

	require.NoError(t, channelwire.WriteChannelMessage(ctx, conn, &leapmuxv1.ChannelMessage{
		ChannelId:  unscopedChannelID,
		Ciphertext: []byte("blocked"),
	}))
	select {
	case msg := <-workerMsgs:
		require.Failf(t, "delegation relay must not forward unscoped channel", "got %v", msg)
	case <-time.After(100 * time.Millisecond):
	}

	require.NoError(t, channelwire.WriteChannelMessage(ctx, conn, &leapmuxv1.ChannelMessage{
		ChannelId:  scopedChannelID,
		Ciphertext: []byte("allowed"),
	}))
	select {
	case msg := <-workerMsgs:
		got := msg.GetChannelMessage()
		require.NotNil(t, got)
		assert.Equal(t, scopedChannelID, got.GetChannelId())
		assert.Equal(t, []byte("allowed"), got.GetCiphertext())
	case <-time.After(time.Second):
		require.Fail(t, "expected scoped delegation channel message to reach worker")
	}
}

// toWorkerRecorder records what the Hub writes to one Worker connection.
type toWorkerRecorder struct {
	mu   sync.Mutex
	sent []*leapmuxv1.ConnectResponse
}

func (r *toWorkerRecorder) write(msg *leapmuxv1.ConnectResponse) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sent = append(r.sent, msg)
	return nil
}

// channelMessages counts the ChannelMessage frames the Worker received.
func (r *toWorkerRecorder) channelMessages() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, msg := range r.sent {
		if msg.GetChannelMessage() != nil {
			n++
		}
	}
	return n
}

// closes returns the channel ids of the ChannelClose frames the Worker
// received, in order.
func (r *toWorkerRecorder) closes() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var ids []string
	for _, msg := range r.sent {
		if c := msg.GetChannelClose(); c != nil {
			ids = append(ids, c.GetChannelId())
		}
	}
	return ids
}

// fromWorker relays one frame of channelID from the Worker to the frontend, as
// the Worker stream's receive loop does.
func fromWorker(ctx context.Context, svc *WorkerConnectorService, conn *workermgr.Conn, workerID, channelID string, ciphertext int) error {
	return svc.processWorkerMessage(ctx, conn, workerID, &leapmuxv1.ConnectRequest{
		Payload: &leapmuxv1.ConnectRequest_ChannelMessageResp{ChannelMessageResp: &leapmuxv1.ChannelMessage{
			ChannelId:  channelID,
			Ciphertext: make([]byte, ciphertext),
		}},
	}, nil)
}

// A channel that floods a tab's relay closes alone, end to end: the Hub
// forgets it, the Worker is told, and the frontend reads its close. The relay
// connection and the tab's other channel on the same Worker keep working.
//
// The shedding frame arrives through RelayWorkerMessage, which holds the
// channel's operation lock, and a close takes that lock. A shed path that
// closed the channel inline would deadlock right here, so the flood runs
// against a deadline instead of hanging the suite.
func TestChannelRelay_OverflowClosesOnlyTheOverflowingChannel(t *testing.T) {
	t.Parallel()

	fx := newDelegationRelayFixture(t)
	cm := channelmgr.New(0)
	wm := workermgr.New(workermgr.DenyAllReach())
	channelA, channelB := id.Generate(), id.Generate()
	cm.RegisterForWorkerConn(channelA, fx.workerID, 0, fx.userID, fx.authInfo, nil)
	cm.RegisterForWorkerConn(channelB, fx.workerID, 0, fx.userID, fx.authInfo, nil)
	toWorker := &toWorkerRecorder{}
	wconn := workermgrtest.NewConnWithWrite(t, fx.workerID, toWorker.write)
	_, _ = wm.Register(wconn)

	const budget = 2 << 20
	pool := sendq.NewPool(sendq.PoolConfig{Capacity: budget, MinFloor: budget, MaxFloor: budget})
	srv := httptest.NewServer(NewChannelRelayHandler(fx.st, hubtestutil.TestSecretHasher(), wm, cm, newTestAuthContexts(t), nil, insecureCookies, pool).WithTokenValidator(fx.tv))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn := fx.dial(ctx, t, srv)
	defer func() { _ = conn.CloseNow() }()
	conn.SetReadLimit(channelwire.WSReadLimit)

	// A channel binds to the connection at its first frame from the frontend.
	for _, channelID := range []string{channelA, channelB} {
		require.NoError(t, channelwire.WriteChannelMessage(ctx, conn, &leapmuxv1.ChannelMessage{
			ChannelId: channelID, Ciphertext: []byte("bind"),
		}))
	}
	require.Eventually(t, func() bool { return toWorker.channelMessages() == 2 }, 30*time.Second, time.Millisecond,
		"precondition: both channels are bound to the connection")

	// The frontend reads nothing, so the Hub's socket fills, and then its
	// queue, until the queue sheds A.
	svc := &WorkerConnectorService{hasher: hubtestutil.TestSecretHasher(), channelMgr: cm}
	flooded := make(chan error, 1)
	go func() {
		for i := uint64(1); i < 20000; i++ {
			if !cm.Exists(channelA) {
				flooded <- nil
				return
			}
			if err := fromWorker(ctx, svc, wconn, fx.workerID, channelA, 32<<10); err != nil {
				flooded <- err
				return
			}
		}
		flooded <- errors.New("the flood never shed the channel")
	}()
	select {
	case err := <-flooded:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal("the flood did not finish: a shed path closed the channel inline and deadlocked")
	}

	assert.False(t, cm.Exists(channelA), "the flooding channel is gone")
	assert.True(t, cm.Exists(channelB), "the other channel stays")
	require.Eventually(t, func() bool { return len(toWorker.closes()) > 0 }, 30*time.Second, time.Millisecond,
		"the Worker must be told that the channel closed")

	// B still relays, and the socket is open: the frontend reads A's frames
	// that left before the shed, then A's close, then B's frame.
	require.NoError(t, fromWorker(ctx, svc, wconn, fx.workerID, channelB, 16))
	require.True(t, cm.Exists(channelB))
	sawClose := false
	for {
		msg, err := channelwire.ReadChannelMessage(ctx, conn)
		require.NoError(t, err, "the relay connection must stay open")
		if msg.GetChannelId() == channelA {
			require.False(t, sawClose, "no frame of the shed channel may follow its close")
			sawClose = channelwire.IsCloseNotification(msg)
			continue
		}
		require.Equal(t, channelB, msg.GetChannelId())
		require.True(t, sawClose, "the frontend reads the shed channel's close before the later frame of B")
		break
	}
	assert.Equal(t, []string{channelA}, toWorker.closes(), "the Worker is told once, and only about A")
}

// A's frame can shed B, while RelayWorkerMessage holds A's operation lock and
// a frontend frame of B holds B's. A shed path that closed B inline would wait
// for B's lock under A's, and the frontend frame would never let go: the
// classic two-lock deadlock. The close of B must wait on its own goroutine.
func TestChannelRelay_OverflowThatShedsAnotherChannelDoesNotDeadlock(t *testing.T) {
	t.Parallel()

	const (
		userID   = "user"
		connID   = "conn"
		workerID = "w1"
		// fillRelayDataBudget fills lane "ch-1", so B is that channel.
		channelA = "ch-2"
		channelB = "ch-1"
	)
	cm := channelmgr.New(0)
	wm := workermgr.New(workermgr.DenyAllReach())
	toWorker := &toWorkerRecorder{}
	wconn := workermgrtest.NewConnWithWrite(t, workerID, toWorker.write)
	_, _ = wm.Register(wconn)
	h := &ChannelRelayHandler{workerMgr: wm, channelMgr: cm, closeDispatcher: newWorkerCloseDispatcher(wm)}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	writer := newRelayWriter(ctx, sendq.NewMaxBytesPoolForTest(), parkForeverWrite, cancel, func(channelID string) {
		h.closeShedChannel(userID, connID, channelID)
	}, endpointChannel, userID, connID)
	cm.BindUser(userID, connID, writer.enqueue, cancel)
	allow := func(channelmgr.ChannelInfo) bool { return true }
	for _, channelID := range []string{channelA, channelB} {
		cm.RegisterForWorkerConn(channelID, workerID, 0, userID, channelmgr.AuthInfo{}, nil)
		_, bound, err := cm.UseAuthorizedChannel(channelID, connID, allow, nil)
		require.NoError(t, err)
		require.True(t, bound)
	}

	// B fills the queue behind a parked drain, so B holds the most.
	parkTheDrain(t, writer)
	fillRelayDataBudget(t, writer)

	// A frontend frame of B holds B's operation lock until released.
	holding, release := make(chan struct{}), make(chan struct{})
	routed := make(chan struct{})
	go func() {
		defer close(routed)
		_, _, _ = cm.UseAuthorizedChannel(channelB, connID, allow, func(channelmgr.ChannelInfo) error {
			close(holding)
			<-release
			return nil
		})
	}()
	<-holding

	svc := &WorkerConnectorService{hasher: hubtestutil.TestSecretHasher(), channelMgr: cm}
	relayed := make(chan error, 1)
	go func() { relayed <- fromWorker(ctx, svc, wconn, workerID, channelA, 16) }()
	select {
	case err := <-relayed:
		require.NoError(t, err, "A's frame is admitted once B is shed")
	case <-time.After(30 * time.Second):
		t.Fatal("A's frame did not return: the shed of B was closed inline under A's lock")
	}
	close(release)
	<-routed

	require.Eventually(t, func() bool { return !cm.Exists(channelB) }, 30*time.Second, time.Millisecond,
		"the shed channel is closed once its lock is free")
	require.Eventually(t, func() bool { return len(toWorker.closes()) == 1 }, 30*time.Second, time.Millisecond)
	assert.Equal(t, []string{channelB}, toWorker.closes())
	assert.True(t, cm.Exists(channelA))
	assert.False(t, writer.inner.IsClosed())
	select {
	case <-ctx.Done():
		t.Fatal("shedding one channel must not tear the connection down")
	default:
	}
}

// The shed belongs to the relay connection whose queue shed the channel. A tab
// that reconnected can rebind the channel to a fresh connection before the
// close of the old connection's shed runs, and that binding is the tab's live
// channel: the close of the old shed must leave it open, and must tell neither
// the fresh connection nor the Worker anything.
func TestChannelRelay_ShedOfAnOldConnectionLeavesAReboundChannelOpen(t *testing.T) {
	t.Parallel()

	const (
		userID    = "user"
		workerID  = "w1"
		channelID = "ch-1"
	)
	cm := channelmgr.New(0)
	wm := workermgr.New(workermgr.DenyAllReach())
	toWorker := &toWorkerRecorder{}
	wconn := workermgrtest.NewConnWithWrite(t, workerID, toWorker.write)
	_, _ = wm.Register(wconn)
	h := &ChannelRelayHandler{workerMgr: wm, channelMgr: cm, closeDispatcher: newWorkerCloseDispatcher(wm)}

	var (
		mu      sync.Mutex
		toFresh []*leapmuxv1.ChannelMessage
	)
	cm.BindUser(userID, "conn-fresh", func(msg *leapmuxv1.ChannelMessage) error {
		mu.Lock()
		defer mu.Unlock()
		toFresh = append(toFresh, msg)
		return nil
	}, func() {})
	cm.RegisterForWorkerConn(channelID, workerID, 0, userID, channelmgr.AuthInfo{}, nil)
	_, bound, err := cm.UseAuthorizedChannel(channelID, "conn-fresh", func(channelmgr.ChannelInfo) bool { return true }, nil)
	require.NoError(t, err)
	require.True(t, bound, "precondition: the channel is bound to the fresh connection")
	freshFrames := func() []*leapmuxv1.ChannelMessage {
		mu.Lock()
		defer mu.Unlock()
		return append([]*leapmuxv1.ChannelMessage(nil), toFresh...)
	}

	h.closeShedChannel(userID, "conn-old", channelID)
	assert.True(t, cm.Exists(channelID), "the shed of the old connection leaves the rebound channel open")
	assert.Empty(t, freshFrames(), "the fresh connection reads no close")

	// The fresh connection's own shed closes the channel. The close of the old
	// shed enqueued nothing, so the Worker hears of the channel exactly once.
	h.closeShedChannel(userID, "conn-fresh", channelID)
	assert.False(t, cm.Exists(channelID))
	frames := freshFrames()
	require.Len(t, frames, 1)
	assert.True(t, channelwire.IsCloseNotification(frames[0]))
	assert.Equal(t, channelID, frames[0].GetChannelId())
	flushCtx, cancelFlush := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancelFlush()
	require.NoError(t, wconn.Flush(flushCtx))
	assert.Equal(t, []string{channelID}, toWorker.closes())
}

// A frame for a channel the Hub does not hold must come back as that channel's
// CLOSE frame. A worker disconnect sends the CLOSE only to the relay connection
// that the channel is bound to, and a channel binds at its first frame. So a
// channel opened just before its worker went away closed with no connection to
// tell. When the tab's relay connected, its frames for that dead channel went
// nowhere, and every request on it waited out the 15-second RPC timeout instead
// of reopening and hearing "worker is offline".
func TestChannelRelay_AnswersAFrameForAnUnknownChannelWithItsClose(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	hubtestutil.CreateTestAdmin(t, st)
	tv, err := auth.NewTokenValidator(st, []byte("0123456789abcdef0123456789abcdef"))
	require.NoError(t, err)
	h := NewChannelRelayHandler(st, hubtestutil.TestSecretHasher(), workermgr.New(workermgr.DenyAllReach()), channelmgr.New(0), newTestAuthContexts(t), nil, insecureCookies, sendq.NewMaxBytesPoolForTest()).
		WithTokenValidator(tv)
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+mintAdminAPIToken(t, st, tv))
	// Generous: the reply arrives in milliseconds, and this only bounds the
	// failure when no reply comes at all.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/ws/channel", &websocket.DialOptions{HTTPHeader: hdr})
	require.NoError(t, err)
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()

	deadChannelID := id.Generate()
	require.NoError(t, channelwire.WriteChannelMessage(ctx, conn, &leapmuxv1.ChannelMessage{
		ChannelId:  deadChannelID,
		Ciphertext: []byte("ping on a channel the Hub already closed"),
	}))

	reply, err := channelwire.ReadChannelMessage(ctx, conn)
	require.NoError(t, err, "a frame for an unknown channel must not go unanswered")
	assert.Equal(t, deadChannelID, reply.GetChannelId())
	assert.Equal(t, leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_CLOSE, reply.GetFlags())
	assert.Empty(t, reply.GetCiphertext())
}

// relayFrontendMessageToWorker owns the four teardown/forward decisions the read
// loop reacts to: a channel with no worker is a no-op; an offline worker or a
// broken worker stream is terminal (the read loop then closes the channel); a
// live worker receives the ciphertext wrapped verbatim.
func TestRelayFrontendMessageToWorker(t *testing.T) {
	t.Parallel()

	msg := func(channelID string) *leapmuxv1.ChannelMessage {
		return &leapmuxv1.ChannelMessage{ChannelId: channelID, Ciphertext: []byte("ct")}
	}
	// The read loop relays a frame inside an operation of its channel.
	withChannels := func(t *testing.T, workerID string, channelIDs ...string) *channelmgr.Manager {
		t.Helper()
		channels := channelmgr.New(0)
		for _, channelID := range channelIDs {
			require.True(t, channels.RegisterForWorkerConn(channelID, workerID, 0, "user", channelmgr.AuthInfo{}, nil))
		}
		return channels
	}

	t.Run("empty worker id is a no-op", func(t *testing.T) {
		h := &ChannelRelayHandler{workerMgr: workermgr.New(workermgr.DenyAllReach()), channelMgr: channelmgr.New(0)}
		err := h.relayFrontendMessageToWorker(channelmgr.ChannelInfo{ChannelID: "ch"}, msg("ch"))
		require.NoError(t, err)
	})

	t.Run("offline worker is terminal", func(t *testing.T) {
		h := &ChannelRelayHandler{workerMgr: workermgr.New(workermgr.DenyAllReach()), channelMgr: withChannels(t, "gone", "ch")}
		err := h.relayFrontendMessageToWorker(
			channelmgr.ChannelInfo{ChannelID: "ch", WorkerID: "gone"}, msg("ch"))
		require.ErrorIs(t, err, errTerminalChannelRelay)
	})

	t.Run("live worker receives the wrapped ciphertext", func(t *testing.T) {
		wm := workermgr.New(workermgr.DenyAllReach())
		var mu sync.Mutex
		var got []*leapmuxv1.ConnectResponse
		conn := workermgrtest.NewConnWithWrite(t, "w1", func(m *leapmuxv1.ConnectResponse) error {
			mu.Lock()
			got = append(got, m)
			mu.Unlock()
			return nil
		})
		_, _ = wm.Register(conn)
		h := &ChannelRelayHandler{workerMgr: wm, channelMgr: withChannels(t, "w1", "ch", "other")}
		err := h.relayFrontendMessageToWorker(
			channelmgr.ChannelInfo{ChannelID: "ch", WorkerID: "w1"}, msg("ch"))
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(got) == 1
		}, time.Second, 5*time.Millisecond)
		mu.Lock()
		defer mu.Unlock()
		assert.Equal(t, "ch", got[0].GetChannelMessage().GetChannelId())
		assert.Equal(t, []byte("ct"), got[0].GetChannelMessage().GetCiphertext())
	})

	t.Run("a shed channel ends that channel only", func(t *testing.T) {
		wm := workermgr.New(workermgr.DenyAllReach())
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		// No pump drains this conn, so its queue fills.
		conn, _ := workermgr.NewConn(ctx, cancel, workermgr.ConnConfig{
			WorkerID:      "w1",
			Pool:          sendq.NewMaxBytesPoolForTest(),
			Write:         func(context.Context, *leapmuxv1.ConnectResponse) error { return nil },
			OnChannelShed: ignoreShedChannel,
			Hello:         workermgrtest.TestHello(),
		})
		t.Cleanup(conn.Fence)
		_, _ = wm.Register(conn)
		h := &ChannelRelayHandler{workerMgr: wm, channelMgr: withChannels(t, "w1", "ch", "other")}

		var err error
		for i := uint64(1); err == nil && i < 2000; i++ {
			err = h.relayFrontendMessageToWorker(channelmgr.ChannelInfo{ChannelID: "ch", WorkerID: "w1"},
				&leapmuxv1.ChannelMessage{ChannelId: "ch", Ciphertext: make([]byte, 60<<10)})
		}
		require.ErrorIs(t, err, errTerminalChannelRelay, "the read loop must close the shed channel")
		select {
		case <-conn.Done():
			t.Fatal("a shed channel must not fence the Worker connection")
		default:
		}
		require.NoError(t, h.relayFrontendMessageToWorker(
			channelmgr.ChannelInfo{ChannelID: "other", WorkerID: "w1"}, msg("other")),
			"the Worker's other channels keep relaying")
	})

	t.Run("fenced worker stream is terminal", func(t *testing.T) {
		wm := workermgr.New(workermgr.DenyAllReach())
		conn := workermgrtest.NewConn(t, "w1")
		_, _ = wm.Register(conn)
		conn.Fence()
		h := &ChannelRelayHandler{workerMgr: wm, channelMgr: channelmgr.New(0)}
		err := h.relayFrontendMessageToWorker(
			channelmgr.ChannelInfo{ChannelID: "ch", WorkerID: "w1"}, msg("ch"))
		require.ErrorIs(t, err, errTerminalChannelRelay)
	})
}

// The cap covers /ws/channel too. It lives in the shared lease registry, so
// this endpoint gets it by construction -- which is exactly why it needs a test
// of its own: the one line here that turns a refusal into a return is the only
// thing standing between a refused registration and a handler that carries on
// serving a socket the registry never indexed.
func TestChannelRelay_RefusesBeyondThePerUserConnectionCap(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	hubtestutil.CreateTestAdmin(t, st)
	tv, err := auth.NewTokenValidator(st, []byte("0123456789abcdef0123456789abcdef"))
	require.NoError(t, err)

	contexts := newTestAuthContexts(t)
	contexts.SetMaxConnectionsPerUser(1)

	h := NewChannelRelayHandler(st, hubtestutil.TestSecretHasher(), workermgr.New(workermgr.DenyAllReach()), channelmgr.New(0),
		contexts, nil, insecureCookies, sendq.NewMaxBytesPoolForTest()).WithTokenValidator(tv)
	bearer := mintAdminAPIToken(t, st, tv)

	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/channel"
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+bearer)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// The account's ONE slot is taken through the registry rather than by
	// dialling a socket and trusting it to bind first.
	//
	// websocket.Dial returns as soon as the server writes the 101 upgrade, which
	// acceptWebSocket does BEFORE bind reaches the registry's lock -- so "dial A, then
	// dial B" does not order A's lease ahead of B's. Deschedule A's handler in
	// that window and B binds first, is granted the only slot, and the socket
	// the assertions then read from is the healthy one: the read blocks to its
	// deadline and reports no close status at all. /ws/userevents can order this
	// because it sends a bootstrap frame a client can wait for; /ws/channel
	// sends nothing on connect, so there is no such barrier to wait on and the
	// precondition has to be established directly.
	admin, err := st.Users().GetByUsername(context.Background(), "admin")
	require.NoError(t, err)
	releaseOccupant, outcome := contexts.RegisterAuthenticatedLease(
		context.Background(),
		&auth.UserInfo{
			ID:         userid.MustNew(admin.ID),
			Credential: auth.SessionCredential("occupant"),
		},
		func() {},
	)
	require.Equal(t, auth.LeaseGranted, outcome,
		"precondition: the account holds its one permitted connection")
	defer releaseOccupant()

	refused, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPHeader: hdr})
	require.NoError(t, err, "the upgrade must succeed -- the refusal is a close code")
	defer func() { _ = refused.Close(websocket.StatusInternalError, "") }()

	_, _, err = refused.Read(ctx)
	require.Error(t, err)
	assert.Equal(t, websocket.StatusPolicyViolation, websocket.CloseStatus(err),
		"a connection past the cap must be closed, not served")

	var closeErr websocket.CloseError
	require.ErrorAs(t, err, &closeErr)
	assert.Equal(t, contracts.CloseReasonTooManyConnections, closeErr.Reason,
		"the same token both endpoints send, so one client mapping covers both")

	// ...and the slot is a slot, not a latch: once the occupant lets go, the
	// next dial is served. Without this the test would still pass if the cap
	// refused every connection unconditionally.
	releaseOccupant()
	admitted, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPHeader: hdr})
	require.NoError(t, err)
	defer func() { _ = admitted.Close(websocket.StatusNormalClosure, "") }()
	readCtx, cancelRead := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancelRead()
	_, _, err = admitted.Read(readCtx)
	assert.Equal(t, -1, int(websocket.CloseStatus(err)),
		"a connection within the cap must be served, not closed")
}

// detachOnRecheck drops the media link during the first auth check after registration.
type detachOnRecheck struct {
	AuthFreshnessChecker
	calls  int
	detach func()
}

func (d *detachOnRecheck) IsAuthContextCurrent(user *auth.UserInfo) bool {
	d.calls++
	if d.calls == 2 {
		d.detach()
	}
	return d.AuthFreshnessChecker.IsAuthContextCurrent(user)
}

func TestMediaChannelRelay_OpenTOCTOUClassEnforcementAndUnregisterByMediaConn(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	hubtestutil.CreateTestAdmin(t, st)
	admin, err := st.Users().GetByUsername(context.Background(), "admin")
	require.NoError(t, err)
	tv, err := auth.NewTokenValidator(st, []byte("0123456789abcdef0123456789abcdef"))
	require.NoError(t, err)
	bearer := mintAdminAPIToken(t, st, tv)

	wMgr := workermgr.New(NewWorkerReachAuthorizer(st))
	cMgr := channelmgr.New(0)
	pending := workermgr.NewPendingRequests(func() time.Duration { return 5 * time.Second })
	contexts := newTestAuthContexts(t)

	// Create an owned worker row so WorkerReachAuthorizer allows admin.
	workerID := "worker-media-test"
	require.NoError(t, st.Workers().Create(context.Background(), store.CreateWorkerParams{
		ID:            workerID,
		AuthTokenHash: hubtestutil.TestSecretHasher().Hash("worker-secret"),
		RegisteredBy:  userid.MustNew(admin.ID),
		PublicKeys:    store.WorkerPublicKeysFromProto(workerkeystest.Keys(workerkeystest.SeededWorkerFill)),
	}))

	ctrlSent := make(chan *leapmuxv1.ConnectResponse, 16)
	ctrlCtx, cancelCtrl := context.WithCancel(context.Background())
	defer cancelCtrl()
	ctrlConn, ctrlPump := workermgr.NewConn(ctrlCtx, cancelCtrl, workermgr.ConnConfig{
		WorkerID:      workerID,
		Owner:         admin.ID,
		Pool:          sendq.NewMaxBytesPoolForTest(),
		Write:         func(_ context.Context, m *leapmuxv1.ConnectResponse) error { ctrlSent <- m; return nil },
		OnChannelShed: func(string) {},
		Hello: &leapmuxv1.WorkerHello{
			EncryptionMode: leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM,
		},
	})
	go func() {
		for {
			select {
			case <-ctrlPump.Ready():
				if err := ctrlPump.DrainTurn(); err != nil {
					return
				}
			case <-ctrlCtx.Done():
				return
			}
		}
	}()
	_, err = wMgr.Register(ctrlConn)
	require.NoError(t, err)
	t.Cleanup(func() { wMgr.Unregister(workerID, ctrlConn) })

	channelSvc := NewChannelService(st, wMgr, cMgr, pending, contexts)

	connectSrv := connect.NewServer()
	leapmuxv1connect.RegisterChannelServiceHandler(connectSrv, channelSvc)
	rpcMux := http.NewServeMux()
	connecthttp.Mount(rpcMux, connectSrv)
	rpcSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := auth.WithUser(r.Context(), &auth.UserInfo{
			ID:         userid.MustNew(admin.ID),
			Scopes:     authscope.UnscopedGrant(),
			Credential: auth.SessionCredential("sess-media"),
		})
		rpcMux.ServeHTTP(w, r.WithContext(ctx))
	}))
	t.Cleanup(rpcSrv.Close)

	rpcClient := leapmuxv1connect.NewChannelServiceClient(connect.NewClient(
		connecthttp.NewTransport(rpcSrv.Client(), rpcSrv.URL, connecthttp.WithReadMaxBytes(0)),
	))
	callOpenMedia := func() (*leapmuxv1.OpenChannelResponse, *connect.Header, error) {
		ctx, info := connect.NewClientContext(context.Background())
		resp, err := rpcClient.OpenChannel(ctx, &leapmuxv1.OpenChannelRequest{
			WorkerId:         workerID,
			HandshakePayload: []byte("hs"),
			ChannelClass:     leapmuxv1.ChannelClass_CHANNEL_CLASS_MEDIA,
		})
		return resp, info.ResponseHeader(), err
	}

	// 1. OpenChannel(MEDIA) before media Conn attaches returns plain CodeUnavailable with NO workerUnreachableMetaKey header.
	_, hdr, err := callOpenMedia()
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnavailable, connect.CodeOf(err))
	assert.Empty(t, hdr.Get(workerUnreachableMetaKey),
		"unavailable media stream must not tag the worker as offline")

	// 2. Attach mediaConn1 and verify media relay routes frames ONLY to mediaConn1, while control relay rejects binding it.
	media1Sent := make(chan *leapmuxv1.ConnectResponse, 16)
	m1Ctx, cancelM1 := context.WithCancel(context.Background())
	defer cancelM1()
	media1, m1Pump := workermgr.NewMediaConn(m1Ctx, cancelM1, workermgr.MediaConnConfig{
		WorkerID:      workerID,
		Owner:         admin.ID,
		Pool:          sendq.NewMaxBytesPoolForTest(),
		Write:         func(_ context.Context, m *leapmuxv1.ConnectResponse) error { media1Sent <- m; return nil },
		OnChannelShed: func(string) {},
	})
	go func() {
		for {
			select {
			case <-m1Pump.Ready():
				if err := m1Pump.DrainTurn(); err != nil {
					return
				}
			case <-m1Ctx.Done():
				return
			}
		}
	}()
	_, err = wMgr.AttachMediaConn(workerID, ctrlConn.ConnID(), media1)
	require.NoError(t, err)

	channelSvc.authFreshness = &detachOnRecheck{
		AuthFreshnessChecker: contexts,
		detach:               func() { wMgr.DetachMediaConn(workerID, ctrlConn.ConnID(), media1) },
	}
	_, hdr, err = callOpenMedia()
	require.ErrorContains(t, err, "disconnected before channel open")
	assert.Equal(t, connect.CodeUnavailable, connect.CodeOf(err))
	assert.Empty(t, hdr.Get(workerUnreachableMetaKey))
	require.Empty(t, ctrlSent)
	_, err = wMgr.AttachMediaConn(workerID, ctrlConn.ConnID(), media1)
	require.NoError(t, err)

	// Register one control channel and one media channel bound to media1 using the
	// same bearer credential that the relay WebSockets authenticate with.
	bearerUser, err := tv.ValidateBearer(context.Background(), bearer)
	require.NoError(t, err)
	bearerAuth := channelAuthInfo(bearerUser)
	require.True(t, cMgr.RegisterForWorkerConnWithClass("ch-ctrl", workerID, ctrlConn.ConnID(), 0, leapmuxv1.ChannelClass_CHANNEL_CLASS_CONTROL, admin.ID, bearerAuth, nil))
	require.True(t, cMgr.RegisterForWorkerConnWithClass("ch-media-1", workerID, ctrlConn.ConnID(), media1.ConnID(), leapmuxv1.ChannelClass_CHANNEL_CLASS_MEDIA, admin.ID, bearerAuth, nil))

	ctrlRelay := NewChannelRelayHandler(st, hubtestutil.TestSecretHasher(), wMgr, cMgr, contexts, nil, insecureCookies, sendq.NewMaxBytesPoolForTest()).
		WithTokenValidator(tv).WithChannelCloseEnqueuer(channelSvc)
	mediaRelay := NewChannelRelayHandlerForClass(st, hubtestutil.TestSecretHasher(), wMgr, cMgr, contexts, nil, insecureCookies, sendq.NewMaxBytesPoolForTest(), leapmuxv1.ChannelClass_CHANNEL_CLASS_MEDIA).
		WithTokenValidator(tv).WithChannelCloseEnqueuer(channelSvc)

	mux := http.NewServeMux()
	mux.Handle(contracts.WSRouteChannel, ctrlRelay)
	mux.Handle(contracts.WSRouteChannelMedia, mediaRelay)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	wsBase := "ws" + strings.TrimPrefix(srv.URL, "http")
	dialHdr := http.Header{"Authorization": []string{"Bearer " + bearer}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ctrlWS, _, err := websocket.Dial(ctx, wsBase+contracts.WSRouteChannel, &websocket.DialOptions{
		HTTPHeader:   dialHdr,
		Subprotocols: []string{contracts.WSSubprotocolChannelRelay},
	})
	require.NoError(t, err)
	defer func() { _ = ctrlWS.CloseNow() }()

	mediaWS, _, err := websocket.Dial(ctx, wsBase+contracts.WSRouteChannelMedia, &websocket.DialOptions{
		HTTPHeader:   dialHdr,
		Subprotocols: []string{contracts.WSSubprotocolChannelMediaRelay},
	})
	require.NoError(t, err)
	defer func() { _ = mediaWS.CloseNow() }()

	// Sending a media channel frame over /ws/channel must be rejected with a close sentinel (cross-class bind refused).
	require.NoError(t, channelwire.WriteChannelMessage(ctx, ctrlWS, &leapmuxv1.ChannelMessage{
		ChannelId:  "ch-media-1",
		Ciphertext: []byte("wrong-socket"),
	}))
	reply, err := channelwire.ReadChannelMessage(ctx, ctrlWS)
	require.NoError(t, err)
	assert.Equal(t, "ch-media-1", reply.GetChannelId())
	assert.True(t, channelwire.IsCloseNotification(reply), "cross-class frame on /ws/channel must receive close sentinel")

	// Sending the media channel frame over /ws/channel-media succeeds and lands on media1 (not ctrlConn).
	require.NoError(t, channelwire.WriteChannelMessage(ctx, mediaWS, &leapmuxv1.ChannelMessage{
		ChannelId:  "ch-media-1",
		Ciphertext: []byte("media-payload"),
	}))
	select {
	case got := <-media1Sent:
		assert.Equal(t, "ch-media-1", got.GetChannelMessage().GetChannelId())
		assert.Equal(t, []byte("media-payload"), got.GetChannelMessage().GetCiphertext())
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for media frame on media1")
	}

	// 3. Replace media1 with media2 and register ch-media-2 on media2; UnregisterByMediaConn(media1)
	// must close ONLY ch-media-1, notify the Worker on ctrlConn, and leave ch-ctrl and ch-media-2 alive.
	m2Ctx, cancelM2 := context.WithCancel(context.Background())
	defer cancelM2()
	media2, _ := workermgr.NewMediaConn(m2Ctx, cancelM2, workermgr.MediaConnConfig{
		WorkerID:      workerID,
		Owner:         admin.ID,
		Pool:          sendq.NewMaxBytesPoolForTest(),
		Write:         func(context.Context, *leapmuxv1.ConnectResponse) error { return nil },
		OnChannelShed: func(string) {},
	})
	replaced, err := wMgr.AttachMediaConn(workerID, ctrlConn.ConnID(), media2)
	require.NoError(t, err)
	assert.Same(t, media1, replaced)

	require.True(t, cMgr.RegisterForWorkerConnWithClass("ch-media-2", workerID, ctrlConn.ConnID(), media2.ConnID(), leapmuxv1.ChannelClass_CHANNEL_CLASS_MEDIA, admin.ID, bearerAuth, nil))

	// Leave the replacement media pump idle. Even when it sheds a channel,
	// the control pump must deliver the close below.
	frame := &leapmuxv1.ConnectResponse{Payload: &leapmuxv1.ConnectResponse_ChannelMessage{
		ChannelMessage: &leapmuxv1.ChannelMessage{ChannelId: "saturated", Ciphertext: make([]byte, 64<<10)},
	}}
	for range sendq.DefaultMaxBytes/(64<<10) + 1 {
		if err = media2.Send(frame); err != nil {
			break
		}
	}
	require.ErrorIs(t, err, workermgr.ErrChannelShed)

	closed := cMgr.UnregisterByMediaConn(workerID, media1.ConnID())
	require.Len(t, closed, 1)
	assert.Equal(t, "ch-media-1", closed[0].ChannelID)
	channelSvc.enqueueChannelCloses(closed)

	assert.True(t, cMgr.Exists("ch-ctrl"), "control channel must survive media1 teardown")
	assert.True(t, cMgr.Exists("ch-media-2"), "replacement media2 channel must survive media1 teardown")
	assert.False(t, cMgr.Exists("ch-media-1"))

	// Control stream must receive ChannelCloseNotification for ch-media-1.
	select {
	case ctrlMsg := <-ctrlSent:
		require.NotNil(t, ctrlMsg.GetChannelClose())
		assert.Equal(t, "ch-media-1", ctrlMsg.GetChannelClose().GetChannelId())
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for ChannelCloseNotification on control stream")
	}
}

func TestMediaRelayRejectsStaleWorkerConnection(t *testing.T) {
	t.Parallel()
	mgr := channelmgr.New(0)
	const class = leapmuxv1.ChannelClass_CHANNEL_CLASS_MEDIA
	require.True(t, mgr.RegisterForWorkerConnWithClass("stream", "worker", 1, 3, class, "user", channelmgr.AuthInfo{}, nil))
	var delivered []string
	mgr.BindUserForClass("user", "viewer", class, func(msg *leapmuxv1.ChannelMessage) error {
		delivered = append(delivered, string(msg.GetCiphertext()))
		return nil
	}, func() {})
	_, bound, err := mgr.UseAuthorizedChannel("stream", "viewer", func(channelmgr.ChannelInfo) bool { return true }, func(channelmgr.ChannelInfo) error { return nil })
	require.NoError(t, err)
	require.True(t, bound)
	handler := &WorkerMediaStreamHandler{connector: &WorkerConnectorService{channelMgr: mgr}}
	send := func(id uint64, data string) {
		require.NoError(t, handler.processMediaMessage("worker", id, &leapmuxv1.ConnectRequest{
			Payload: &leapmuxv1.ConnectRequest_ChannelMessageResp{ChannelMessageResp: &leapmuxv1.ChannelMessage{ChannelId: "stream", Ciphertext: []byte(data)}},
		}))
	}
	send(2, "stale")
	send(3, "current")
	assert.Equal(t, []string{"current"}, delivered)
}

// A close always races with the frames that the Worker already sent, so those
// frames are ordinary. A frame for a live channel of another connection is not.
//
// Not parallel: it captures the default logger.
func TestMediaRelayWarnsOnlyForAFrameOfALiveForeignChannel(t *testing.T) {
	logged := testutil.CaptureDefaultLogger(t)
	mgr := channelmgr.New(0)
	const class = leapmuxv1.ChannelClass_CHANNEL_CLASS_MEDIA
	handler := &WorkerMediaStreamHandler{connector: &WorkerConnectorService{channelMgr: mgr}}
	send := func(mediaConnID uint64) {
		require.NoError(t, handler.processMediaMessage("worker", mediaConnID, &leapmuxv1.ConnectRequest{
			Payload: &leapmuxv1.ConnectRequest_ChannelMessageResp{ChannelMessageResp: &leapmuxv1.ChannelMessage{ChannelId: "stream", Ciphertext: []byte("frame")}},
		}))
	}
	warnings := func() int { return strings.Count(logged.String(), "level=WARN") }
	require.True(t, mgr.RegisterForWorkerConnWithClass("stream", "worker", 1, 3, class, "user", channelmgr.AuthInfo{}, nil))
	mgr.BindUserForClass("user", "viewer", class, func(*leapmuxv1.ChannelMessage) error { return nil }, func() {})
	_, bound, err := mgr.UseAuthorizedChannel("stream", "viewer", func(channelmgr.ChannelInfo) bool { return true }, func(channelmgr.ChannelInfo) error { return nil })
	require.NoError(t, err)
	require.True(t, bound)

	send(2)
	assert.Equal(t, 1, warnings(), "a frame from a media connection that does not own the channel must warn")

	require.Len(t, mgr.UnbindUserAndCleanup("user", "viewer"), 1)
	logged.Reset()
	for range 8 {
		send(3)
	}
	assert.Zero(t, warnings(), "the frames in flight after a viewer left are ordinary")
	assert.Equal(t, 8, strings.Count(logged.String(), "level=DEBUG"))
}
