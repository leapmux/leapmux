package controlipc_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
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

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/hubtransport/hubtransporttest"
	"github.com/leapmux/leapmux/internal/hubrpc"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
)

// These cases cover the reported failure directly: inside a spawned agent,
// `leapmux control tab list`, `worker list` and `agent send` all died with
// "http2: unencrypted HTTP/2 not enabled" against a plaintext hub, while
// `whoami` -- which the worker answers itself -- kept working.
//
// Every hub-bound call from a spawned agent goes through one of the two types
// here, so a plaintext hub and an HTTP/1.1-only hub are both exercised end to
// end, over the real wire protocol.

const testBearer = "delegation-bearer-for-u-1"

// stubDelegation supplies the per-user bearer the bridges present upstream.
type stubDelegation struct{ err error }

func (s stubDelegation) GetBearer(context.Context, userid.UserID) (string, error) {
	if s.err != nil {
		return "", s.err
	}
	return testBearer, nil
}

func (stubDelegation) DropBearer(context.Context, userid.UserID, string) error { return nil }

// rotatingDelegation hands out "fenced" until a caller drops it, and "fresh"
// after that. It records each drop.
type rotatingDelegation struct {
	mu      sync.Mutex
	dropped []string
}

func (d *rotatingDelegation) GetBearer(context.Context, userid.UserID) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.dropped) > 0 {
		return "fresh", nil
	}
	return "fenced", nil
}

func (d *rotatingDelegation) DropBearer(_ context.Context, _ userid.UserID, bearer string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.dropped = append(d.dropped, bearer)
	return nil
}

func (d *rotatingDelegation) drops() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.dropped...)
}

// fakeWorkspaceService answers ListTabs and records the credential and the
// HTTP version it saw.
//
// gotProto records `r.Proto` and NOT `req.Peer().Protocol`, the way
// userEventsHandler does. Peer().Protocol is the RPC protocol token
// ("grpc"/"connect"), which reads the same against an h2c hub and an
// HTTP/1.1-only one -- so it cannot tell whether the unary lane took the h2c
// preference this package exists to provide.
type fakeWorkspaceService struct {
	leapmuxv1connect.UnimplementedWorkspaceServiceHandler
	gotAuth  string
	gotProto string
	// refused is a credential that ListTabs refuses as the hub refuses a
	// revoked token. Empty refuses none.
	refused string
}

func (f *fakeWorkspaceService) ListTabs(ctx context.Context, req *leapmuxv1.ListTabsRequest) (*leapmuxv1.ListTabsResponse, error) {
	info, _ := connect.CallInfoForServerContext(ctx)
	f.gotAuth = info.RequestHeader().Get("Authorization")
	if f.refused != "" && f.gotAuth == f.refused {
		return nil, connect.NewError(connect.CodeUnauthenticated, "unauthenticated: token revoked")
	}
	if proto, ok := requestProtoFrom(ctx); ok {
		f.gotProto = proto
	}
	return &leapmuxv1.ListTabsResponse{
		Tabs: []*leapmuxv1.WorkspaceTab{{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "t-1"}}},
	}, nil
}

// requestProtoKey carries the HTTP version down to the handler. ConnectRPC
// hands a handler no *http.Request, and Peer().Protocol answers a different
// question, so the surrounding mux records it.
type requestProtoKey struct{}

func requestProtoFrom(ctx context.Context) (string, bool) {
	proto, ok := ctx.Value(requestProtoKey{}).(string)
	return proto, ok
}

// recordRequestProto wraps a handler so the request's HTTP version reaches it.
func recordRequestProto(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestProtoKey{}, r.Proto)))
	})
}

// userEventsHandler serves /ws/userevents: it records the credential from the
// upgrade and writes one length-prefixed WatchUserEvent.
type userEventsHandler struct {
	gotAuth  chan string
	gotProto chan string
	gotQuery chan url.Values
	// refused is a credential that the upgrade refuses with 401, as the hub
	// refuses a revoked token. Empty refuses none.
	refused string
}

func newUserEventsHandler() *userEventsHandler {
	return &userEventsHandler{
		gotAuth:  make(chan string, 1),
		gotProto: make(chan string, 1),
		gotQuery: make(chan url.Values, 1),
	}
}

func (h *userEventsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	select {
	case h.gotAuth <- r.Header.Get("Authorization"):
	default:
	}
	select {
	case h.gotProto <- r.Proto:
	default:
	}
	select {
	case h.gotQuery <- r.URL.Query():
	default:
	}
	if h.refused != "" && r.Header.Get("Authorization") == h.refused {
		http.Error(w, "unauthenticated: token revoked", http.StatusUnauthorized)
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols: []string{contracts.WSSubprotocolUserEventsRelay},
	})
	if err != nil {
		return
	}
	defer func() { _ = conn.Close(websocket.StatusInternalError, "") }()

	event, err := proto.Marshal(&leapmuxv1.WatchUserEvent{})
	if err != nil {
		return
	}
	if err := channelwire.WriteFramedBytes(r.Context(), conn, event); err != nil {
		return
	}
	_ = conn.Close(websocket.StatusNormalClosure, "")
}

// startHub serves the WorkspaceService and /ws/userevents on one listener,
// the way the real hub does. newServer picks the protocols it offers.
func startHub(t *testing.T, newServer func(*testing.T, http.Handler) *httptest.Server) (string, *fakeWorkspaceService, *userEventsHandler) {
	t.Helper()
	workspaces := &fakeWorkspaceService{}
	events := newUserEventsHandler()
	mux := http.NewServeMux()
	connectServer := connect.NewServer()
	leapmuxv1connect.RegisterWorkspaceServiceHandler(connectServer, workspaces)
	connecthttp.Mount(mux, connectServer, connecthttp.WithReadMaxBytes(0))
	mux.Handle(contracts.WSRouteUserEvents, events)
	// The unary handler is wrapped so it sees the request's HTTP version; the
	// WebSocket handler reads r.Proto itself.
	return newServer(t, recordRequestProto(mux)).URL, workspaces, events
}

func mustEndpoint(t *testing.T, url string) *hubtransport.Endpoint {
	t.Helper()
	endpoint, err := hubtransport.New(url)
	require.NoError(t, err)
	t.Cleanup(endpoint.CloseIdleConnections)
	return endpoint
}

// TestHubUnaryBridge_ReachesAPlaintextHub is THE regression test for the
// reported bug. Before the fix, CallHub failed with "http2: unencrypted
// HTTP/2 not enabled" before a single byte reached the network.
func TestHubUnaryBridge_ReachesAPlaintextHub(t *testing.T) {
	hubURL, workspaces, _ := startHub(t, hubtransporttest.NewServer)
	bridge := controlipc.NewHubUnaryBridge(mustEndpoint(t, hubURL), stubDelegation{})

	payload, err := proto.Marshal(&leapmuxv1.ListTabsRequest{})
	require.NoError(t, err)
	out, err := bridge.CallHub(context.Background(), userid.MustNew("u-1"), leapmuxv1connect.WorkspaceServiceListTabsProcedure, payload)
	require.NoError(t, err)

	var resp leapmuxv1.ListTabsResponse
	require.NoError(t, proto.Unmarshal(out, &resp))
	require.Len(t, resp.GetTabs(), 1)
	assert.Equal(t, "t-1", resp.GetTabs()[0].GetTab().GetTabId())
	assert.Equal(t, "Bearer "+testBearer, workspaces.gotAuth, "the delegation bearer must reach the hub")
	// The h2c PREFERENCE, which is the whole reason this lane exists: against a
	// hub that speaks it, the unary call must arrive over HTTP/2 and not fall
	// back. Peer().Protocol answers "connect" for both hubs and cannot say this.
	assert.Equal(t, "HTTP/2.0", workspaces.gotProto, "a hub that speaks h2c must be reached over h2c")
}

// The hub refuses a token that a change to its user's privileges fenced. The
// bridge must drop that token and send the call once more with a new one.
func TestHubUnaryBridge_MintsAgainAfterTheHubRefusesTheToken(t *testing.T) {
	hubURL, workspaces, _ := startHub(t, hubtransporttest.NewServer)
	workspaces.refused = "Bearer fenced"
	delegation := &rotatingDelegation{}
	bridge := controlipc.NewHubUnaryBridge(mustEndpoint(t, hubURL), delegation)

	payload, err := proto.Marshal(&leapmuxv1.ListTabsRequest{})
	require.NoError(t, err)
	out, err := bridge.CallHub(context.Background(), userid.MustNew("u-1"), leapmuxv1connect.WorkspaceServiceListTabsProcedure, payload)

	require.NoError(t, err)
	var resp leapmuxv1.ListTabsResponse
	require.NoError(t, proto.Unmarshal(out, &resp))
	assert.Len(t, resp.GetTabs(), 1)
	assert.Equal(t, "Bearer fresh", workspaces.gotAuth)
	assert.Equal(t, []string{"fenced"}, delegation.drops())
}

// The user event stream of a tab presents the token at its upgrade, and must
// recover from a refused token as a unary call does.
func TestHubEventStreamer_MintsAgainAfterTheHubRefusesTheToken(t *testing.T) {
	hubURL, _, events := startHub(t, hubtransporttest.NewServer)
	events.refused = "Bearer fenced"
	events.gotAuth = make(chan string, 2)
	delegation := &rotatingDelegation{}
	streamer := controlipc.NewHubEventStreamer(mustEndpoint(t, hubURL), delegation)
	payload, err := proto.Marshal(&leapmuxv1.WatchUserRequest{})
	require.NoError(t, err)

	frames := 0
	err = streamer.StreamHub(testutil.DeadlineContext(t), userid.MustNew("u-1"), hubrpc.WatchUserStream, payload, func([]byte) error {
		frames++
		return nil
	})

	require.NoError(t, err)
	assert.Equal(t, 1, frames)
	assert.Equal(t, "Bearer fenced", <-events.gotAuth)
	assert.Equal(t, "Bearer fresh", <-events.gotAuth)
	assert.Equal(t, []string{"fenced"}, delegation.drops())
}

// TestHubUnaryBridge_ReachesAnHTTP11OnlyHub covers the same call against a
// hub behind a reverse proxy with no h2c: the lane falls back rather than
// failing, because a unary Connect call works over HTTP/1.1.
func TestHubUnaryBridge_ReachesAnHTTP11OnlyHub(t *testing.T) {
	hubURL, workspaces, _ := startHub(t, hubtransporttest.NewHTTP1Server)
	bridge := controlipc.NewHubUnaryBridge(mustEndpoint(t, hubURL), stubDelegation{})

	payload, err := proto.Marshal(&leapmuxv1.ListTabsRequest{})
	require.NoError(t, err)
	_, err = bridge.CallHub(context.Background(), userid.MustNew("u-1"), leapmuxv1connect.WorkspaceServiceListTabsProcedure, payload)
	require.NoError(t, err)
	assert.Equal(t, "Bearer "+testBearer, workspaces.gotAuth)
	assert.Equal(t, "HTTP/1.1", workspaces.gotProto, "the fallback is the point of this case")
}

// TestHubEventStreamer_ReachesAPlaintextHub covers the streaming half. It
// failed for a second reason: the streamer shared the unary client, and a
// WebSocket upgrade cannot ride an HTTP/2 connection at all -- so `WatchUser`
// was broken against every remote hub, `https://` included.
func TestHubEventStreamer_ReachesAPlaintextHub(t *testing.T) {
	for name, newServer := range map[string]func(*testing.T, http.Handler) *httptest.Server{
		"h2c hub":           hubtransporttest.NewServer,
		"HTTP/1.1-only hub": hubtransporttest.NewHTTP1Server,
	} {
		t.Run(name, func(t *testing.T) {
			hubURL, _, events := startHub(t, newServer)
			streamer := controlipc.NewHubEventStreamer(mustEndpoint(t, hubURL), stubDelegation{})

			payload, err := proto.Marshal(&leapmuxv1.WatchUserRequest{})
			require.NoError(t, err)

			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()

			frames := make(chan []byte, 4)
			err = streamer.StreamHub(ctx, userid.MustNew("u-1"), hubrpc.WatchUserStream, payload, func(p []byte) error {
				frames <- append([]byte(nil), p...)
				return nil
			})
			require.NoError(t, err)

			require.Len(t, frames, 1)
			// The payload reaches the consumer with the 4-byte length prefix
			// already stripped, so it unmarshals as the event itself.
			var event leapmuxv1.WatchUserEvent
			require.NoError(t, proto.Unmarshal(<-frames, &event))

			assert.Equal(t, "Bearer "+testBearer, <-events.gotAuth, "the upgrade must carry the delegation bearer")
			assert.Equal(t, "HTTP/1.1", <-events.gotProto, "a WebSocket upgrade cannot ride HTTP/2")
		})
	}
}

// Both bridges address a hub method by its full procedure path, as
// hubrpc.Registry keys it. A bare method name is not an address, so each
// bridge refuses it before it mints a bearer or reaches the network.
func TestHubBridges_RefuseABareMethodName(t *testing.T) {
	endpoint := mustEndpoint(t, "http://hub.invalid:4327")

	_, err := controlipc.NewHubUnaryBridge(endpoint, stubDelegation{}).CallHub(context.Background(), userid.MustNew("u-1"), "ListTabs", nil)
	require.ErrorContains(t, err, "hub method not implemented: ListTabs")

	err = controlipc.NewHubEventStreamer(endpoint, stubDelegation{}).StreamHub(context.Background(), userid.MustNew("u-1"), "WatchUser", nil,
		func([]byte) error { t.Error("a refused stream delivers nothing"); return nil })
	require.ErrorContains(t, err, "hub stream method not implemented: WatchUser")
}

// TestHubBridgesDoNotShareOneClient pins the split that the two lanes need.
//
// One shared client is what the bug was: the WebSocket lane forced an HTTP/2
// transport onto the unary lane, and neither lane could hold the timeout it
// needs -- a unary call must have one so a silent hub cannot hang an agent's
// `tab list` for ever, and a subscription must NOT, because the client timeout
// covers the body read and would end the stream on a clock.
func TestHubBridgesDoNotShareOneClient(t *testing.T) {
	endpoint := mustEndpoint(t, "http://hub.invalid:4327")
	bridge := controlipc.NewHubUnaryBridge(endpoint, stubDelegation{})
	streamer := controlipc.NewHubEventStreamer(endpoint, stubDelegation{})

	assert.NotSame(t, bridge.HTTPClient, streamer.HTTPClient)
	assert.NotZero(t, bridge.HTTPClient.Timeout, "a unary hub call must be bounded")
	assert.Zero(t, streamer.HTTPClient.Timeout, "a subscription must not be bounded by a client timeout")
	assert.Equal(t, endpoint.BaseURL(), bridge.ConnectURL)
	assert.Equal(t, endpoint.BaseURL(), streamer.ConnectURL)
}

func TestHubEventStreamer_ForwardsTopicsAndLayoutCursor(t *testing.T) {
	hubURL, _, events := startHub(t, hubtransporttest.NewHTTP1Server)
	streamer := controlipc.NewHubEventStreamer(mustEndpoint(t, hubURL), stubDelegation{})

	wantCursor := []byte{0x01, 0x02, 0xfe, 0xff}
	payload, err := proto.Marshal(&leapmuxv1.WatchUserRequest{
		WorkspaceIds: []string{"ws-a", "ws-b"},
		Topics: []leapmuxv1.UserEventTopic{
			leapmuxv1.UserEventTopic_USER_EVENT_TOPIC_WORKERS,
			leapmuxv1.UserEventTopic_USER_EVENT_TOPIC_LAYOUT_JOURNAL,
		},
		LayoutWorkspaceId: "ws-layout",
		LayoutAfterCursor: wantCursor,
		ClientId:          "cli-tab-1",
	})
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
	defer cancel()
	err = streamer.StreamHub(ctx, userid.MustNew("u-1"), hubrpc.WatchUserStream, payload, func([]byte) error {
		return nil
	})
	require.NoError(t, err)

	q := <-events.gotQuery
	topics, err := channelwire.ParseUserEventsTopicsFromQuery(q)
	require.NoError(t, err)
	assert.Equal(t, []leapmuxv1.UserEventTopic{
		leapmuxv1.UserEventTopic_USER_EVENT_TOPIC_WORKERS,
		leapmuxv1.UserEventTopic_USER_EVENT_TOPIC_LAYOUT_JOURNAL,
	}, topics)
	assert.Equal(t, "ws-layout", channelwire.ParseLayoutWorkspaceIDFromQuery(q))
	gotCursor, err := channelwire.ParseLayoutCursorFromQuery(q)
	require.NoError(t, err)
	assert.Equal(t, wantCursor, gotCursor)
	assert.Equal(t, "ws-a,ws-b", q.Get(contracts.WSParamWorkspaceIDs))
	assert.Equal(t, "cli-tab-1", q.Get(contracts.WSParamClientID))
}

func TestHubEventStreamer_PropagatesConnectCodesForCloseAndHandshakeErrors(t *testing.T) {
	t.Run("WebSocket close errors map to Connect codes", func(t *testing.T) {
		cases := []struct {
			name        string
			closeStatus websocket.StatusCode
			closeReason string
			wantCode    connect.Code
			wantMsgPart string
		}{
			{
				name:        "too_many_connections",
				closeStatus: websocket.StatusPolicyViolation,
				closeReason: contracts.CloseReasonTooManyConnections,
				wantCode:    connect.CodeUnavailable,
				wantMsgPart: "too many open connections",
			},
			{
				name:        "not_found policy close",
				closeStatus: websocket.StatusPolicyViolation,
				closeReason: channelwire.FormatUserEventsPolicyCloseReason("not_found", "workspace ws-missing not found"),
				wantCode:    connect.CodeNotFound,
				wantMsgPart: "workspace ws-missing not found",
			},
			{
				name:        "failed_precondition policy close",
				closeStatus: websocket.StatusPolicyViolation,
				closeReason: channelwire.FormatUserEventsPolicyCloseReason("failed_precondition", "layout cursor out of range"),
				wantCode:    connect.CodeFailedPrecondition,
				wantMsgPart: "layout cursor out of range",
			},
			{
				name:        "invalid_argument policy close",
				closeStatus: websocket.StatusPolicyViolation,
				closeReason: channelwire.FormatUserEventsPolicyCloseReason("invalid_argument", "bad cursor"),
				wantCode:    connect.CodeInvalidArgument,
				wantMsgPart: "bad cursor",
			},
			{
				name:        "permission_denied policy close",
				closeStatus: websocket.StatusPolicyViolation,
				closeReason: channelwire.FormatUserEventsPolicyCloseReason("permission_denied", "forbidden scope"),
				wantCode:    connect.CodePermissionDenied,
				wantMsgPart: "forbidden scope",
			},
			{
				name:        "forbidden close token",
				closeStatus: websocket.StatusPolicyViolation,
				closeReason: contracts.CloseReasonForbidden,
				wantCode:    connect.CodePermissionDenied,
				wantMsgPart: "permission denied",
			},
			{
				name:        "StatusTryAgainLater",
				closeStatus: websocket.StatusTryAgainLater,
				closeReason: "temporarily unavailable, retry",
				wantCode:    connect.CodeUnavailable,
				wantMsgPart: "temporarily unavailable",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				srv := hubtransporttest.NewHTTP1Server(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
						Subprotocols: []string{contracts.WSSubprotocolUserEventsRelay},
					})
					if err != nil {
						return
					}
					_ = conn.Close(tc.closeStatus, tc.closeReason)
				}))
				streamer := controlipc.NewHubEventStreamer(mustEndpoint(t, srv.URL), stubDelegation{})
				payload, err := proto.Marshal(&leapmuxv1.WatchUserRequest{})
				require.NoError(t, err)

				ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
				defer cancel()
				err = streamer.StreamHub(ctx, userid.MustNew("u-1"), hubrpc.WatchUserStream, payload, func([]byte) error {
					return nil
				})
				require.Error(t, err)
				assert.Equal(t, tc.wantCode, connect.CodeOf(err))
				assert.Contains(t, err.Error(), tc.wantMsgPart)
			})
		}
	})

	t.Run("HTTP handshake refusals map to Connect codes", func(t *testing.T) {
		cases := []struct {
			name     string
			status   int
			body     string
			wantCode connect.Code
		}{
			{name: "HTTP 400", status: http.StatusBadRequest, body: "unknown topic", wantCode: connect.CodeInvalidArgument},
			{name: "HTTP 401", status: http.StatusUnauthorized, body: "invalid bearer", wantCode: connect.CodeUnauthenticated},
			{name: "HTTP 403", status: http.StatusForbidden, body: "missing scope", wantCode: connect.CodePermissionDenied},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				srv := hubtransporttest.NewHTTP1Server(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					http.Error(w, tc.body, tc.status)
				}))
				streamer := controlipc.NewHubEventStreamer(mustEndpoint(t, srv.URL), stubDelegation{})
				payload, err := proto.Marshal(&leapmuxv1.WatchUserRequest{})
				require.NoError(t, err)

				ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
				defer cancel()
				err = streamer.StreamHub(ctx, userid.MustNew("u-1"), hubrpc.WatchUserStream, payload, func([]byte) error {
					return nil
				})
				require.Error(t, err)
				assert.Equal(t, tc.wantCode, connect.CodeOf(err))
				assert.Contains(t, err.Error(), tc.body)
			})
		}
	})

	t.Run("invalid topic fails with CodeInvalidArgument without hitting upstream Hub", func(t *testing.T) {
		var hits atomic.Int32
		srv := hubtransporttest.NewHTTP1Server(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			http.Error(w, "should not be dialed", http.StatusBadRequest)
		}))
		streamer := controlipc.NewHubEventStreamer(mustEndpoint(t, srv.URL), stubDelegation{})
		payload, err := proto.Marshal(&leapmuxv1.WatchUserRequest{
			Topics: []leapmuxv1.UserEventTopic{leapmuxv1.UserEventTopic_USER_EVENT_TOPIC_UNSPECIFIED},
		})
		require.NoError(t, err)

		ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
		defer cancel()
		err = streamer.StreamHub(ctx, userid.MustNew("u-1"), hubrpc.WatchUserStream, payload, func([]byte) error {
			return nil
		})
		require.Error(t, err)
		assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
		assert.Zero(t, hits.Load(), "invalid topic must be rejected before dialing the upstream Hub")
	})
}

func TestHubEventStreamer_PropagatesUnclassifiedCloseAndCallbackErrors(t *testing.T) {
	t.Run("StatusInternalError close returns the close error without mapping to nil or Connect", func(t *testing.T) {
		srv := hubtransporttest.NewHTTP1Server(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
				Subprotocols: []string{contracts.WSSubprotocolUserEventsRelay},
			})
			if err != nil {
				return
			}
			_ = conn.Close(websocket.StatusInternalError, "hub internal failure")
		}))
		streamer := controlipc.NewHubEventStreamer(mustEndpoint(t, srv.URL), stubDelegation{})
		payload, err := proto.Marshal(&leapmuxv1.WatchUserRequest{})
		require.NoError(t, err)

		ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
		defer cancel()
		err = streamer.StreamHub(ctx, userid.MustNew("u-1"), hubrpc.WatchUserStream, payload, func([]byte) error {
			return nil
		})
		require.Error(t, err)

		var closeErr websocket.CloseError
		require.ErrorAs(t, err, &closeErr)
		assert.Equal(t, websocket.StatusInternalError, closeErr.Code)
		assert.Equal(t, "hub internal failure", closeErr.Reason)

		var connectErr *connect.Error
		assert.False(t, errors.As(err, &connectErr), "unclassified WebSocket close must not be wrapped as a Connect error")
	})

	t.Run("onPayload sentinel error returns unchanged without mapping to nil or Connect", func(t *testing.T) {
		hubURL, _, _ := startHub(t, hubtransporttest.NewHTTP1Server)
		streamer := controlipc.NewHubEventStreamer(mustEndpoint(t, hubURL), stubDelegation{})
		payload, err := proto.Marshal(&leapmuxv1.WatchUserRequest{})
		require.NoError(t, err)

		sentinelErr := errors.New("consumer stopped reading")
		ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
		defer cancel()
		err = streamer.StreamHub(ctx, userid.MustNew("u-1"), hubrpc.WatchUserStream, payload, func([]byte) error {
			return sentinelErr
		})
		require.ErrorIs(t, err, sentinelErr)

		var connectErr *connect.Error
		assert.False(t, errors.As(err, &connectErr), "onPayload error must not be mapped to a Connect error")
	})
}
